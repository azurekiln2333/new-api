import { useQuery } from '@tanstack/react-query'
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
import { Pencil, Trash2 } from 'lucide-react'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { RowIconActions } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { getNodeUpdateTargets } from '@/features/system-info/api'
import { usePollingVisibility } from '@/hooks/use-polling-visibility'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  type EgressEndpoint,
  type EgressEndpointTestResult,
  type EgressGroup,
  EgressIdError,
  testEgressEndpoint,
} from '../egress-api'
import { useProxySession } from '../hooks/use-proxy-session'
import {
  egressFailureText,
  egressGroupOnlineCount,
  egressNodeOffline,
} from '../lib/egress-display'
import { EgressBulkDomainDialog } from './egress-bulk-domain-dialog'
import { useEgressCatalog } from './egress-catalog-select'
import { DeleteEgressGroupDialog } from './egress-delete-dialog'
import { EgressEndpointsPanel } from './egress-endpoints'
import {
  EgressGroupMutateDialog,
  type EgressConflictState,
} from './egress-group-mutate-dialog'

/**
 * Region groups and egress nodes inside the Proxies "IP / Egress" tab. The
 * node table follows the system-info instance list (API order) and refreshes
 * every 10 seconds while the page is visible; region groups render below it
 * as a card grid.
 */
export function EgressManagement() {
  const { t } = useTranslation()
  const session = useProxySession()
  // Poll only while the egress tab is on screen and the browser tab is
  // visible: switching to Proxies/Subscriptions or hiding the page stops the
  // 10-second refresh; showing it again resumes without remounting.
  const pollingVisibility = usePollingVisibility<HTMLDivElement>()
  const catalog = useEgressCatalog(true, {
    pollInterval: 10_000,
    visible: pollingVisibility.visible,
  })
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
  const [testingIds, setTestingIds] = useState<ReadonlySet<string>>(new Set())
  const [testingBatch, setTestingBatch] = useState(false)
  const [testErrors, setTestErrors] = useState<Record<string, string>>({})
  const [bulkEditing, setBulkEditing] = useState(false)
  const [notice, setNotice] = useState<string | null>(null)
  // The egress rows share the system-instance identity: the instance list
  // reports which node this browser is and which node is the master, so the
  // rows tag Local / Master exactly like the system-info page.
  const selfTargets = useQuery({
    queryKey: ['system-info', 'node-update', 'targets'],
    queryFn: getNodeUpdateTargets,
    staleTime: 30_000,
    retry: false,
    meta: { errorToast: false },
  })
  const selfNodeName = selfTargets.data?.data?.self ?? ''
  const conflictRefreshSeq = useRef(0)
  const groupSentRevision = useRef<number | undefined>(undefined)
  const deleteSentRevision = useRef<number | undefined>(undefined)
  const groupDialogSeq = useRef(0)
  const deleteDialogSeq = useRef(0)

  const refresh = () => {
    void catalog.refetch()
  }

  const handleConflict = (
    groupId: string,
    isCurrent: () => boolean,
    sentRevision?: number
  ): Promise<EgressConflictState> => {
    const seq = ++conflictRefreshSeq.current
    return catalog.refetch().then((result) => {
      if (seq !== conflictRefreshSeq.current || !isCurrent()) {
        return { status: 'idle' as const, seq }
      }
      if (!result.ok) return { status: 'failed' as const, seq }
      const latest = result.groups.find((group) => group.id === groupId)
      if (!latest) return { status: 'deleted' as const, seq }
      if (sentRevision !== undefined && latest.revision === sentRevision) {
        return { status: 'rejected' as const, seq, revision: latest.revision }
      }
      return { status: 'ready' as const, seq }
    })
  }

  const runEndpointTest = async (endpoint: EgressEndpoint) => {
    if (testingIds.has(endpoint.id) || testingBatch) return
    setTestingIds((previous) => new Set(previous).add(endpoint.id))
    setTestErrors((previous) => {
      if (!(endpoint.id in previous)) return previous
      const copy = { ...previous }
      delete copy[endpoint.id]
      return copy
    })
    try {
      const request = session.beginRequest()
      try {
        const result = await testEgressEndpoint(
          endpoint.id,
          undefined,
          request.signal
        )
        if (!session.isCurrent()) return
        if (!result.eligible) {
          const reason = testFailureReason(result, t)
          setTestErrors((previous) => ({
            ...previous,
            [endpoint.id]: reason,
          }))
          setNotice(t('Test failed: {{reason}}', { reason }))
        } else {
          setNotice(t('Endpoint reachable'))
        }
        refresh()
      } finally {
        request.finish()
      }
    } catch (caught: unknown) {
      const message =
        caught instanceof EgressIdError
          ? t('Egress ID exceeds the safe integer range')
          : getServerErrorMessage(caught, t('Operation failed'))
      setTestErrors((previous) => ({ ...previous, [endpoint.id]: message }))
      setNotice(message)
    } finally {
      setTestingIds((previous) => {
        const next = new Set(previous)
        next.delete(endpoint.id)
        return next
      })
    }
  }
  const runAllEndpointTests = async () => {
    if (testingBatch || testingIds.size > 0) return
    const targets = catalog.endpoints.filter((endpoint) => endpoint.enabled)
    if (targets.length === 0) return
    setTestingBatch(true)
    setNotice(null)
    const errors: Record<string, string> = {}
    for (const endpoint of targets) {
      if (!session.isCurrent()) return
      try {
        const request = session.beginRequest()
        try {
          const result = await testEgressEndpoint(
            endpoint.id,
            undefined,
            request.signal
          )
          if (!session.isCurrent()) return
          if (!result.eligible) {
            errors[endpoint.id] = testFailureReason(result, t)
          }
        } finally {
          request.finish()
        }
      } catch (caught: unknown) {
        errors[endpoint.id] =
          caught instanceof EgressIdError
            ? t('Egress ID exceeds the safe integer range')
            : getServerErrorMessage(caught, t('Operation failed'))
      }
    }
    setTestErrors(errors)
    setTestingBatch(false)
    refresh()
  }

  return (
    <div
      ref={pollingVisibility.ref}
      className='flex min-h-0 min-w-0 flex-1 flex-col gap-3 overflow-x-clip overflow-y-auto'
    >
      {notice && (
        <p
          role='status'
          className='text-muted-foreground shrink-0 px-1 text-sm'
        >
          {notice}
        </p>
      )}
      <EgressEndpointsPanel
        endpoints={catalog.endpoints}
        selfNodeName={selfNodeName}
        isPending={catalog.isLoading}
        isError={catalog.isError}
        error={catalog.error}
        isIncomplete={catalog.isIncomplete}
        loaded={catalog.loaded}
        groupNames={
          new Map(catalog.groups.map((group) => [group.id, group.name]))
        }
        onRetry={refresh}
        testingIds={testingIds}
        testErrors={testErrors}
        testingBatch={testingBatch}
        onTest={(endpoint) => void runEndpointTest(endpoint)}
        onTestAll={() => void runAllEndpointTests()}
        onBulkEditDomains={() => setBulkEditing(true)}
        onDomainSaved={(_endpoint, domain) => {
          setNotice(
            domain
              ? t('Domain saved: {{domain}}', { domain })
              : t('Domain cleared')
          )
          refresh()
        }}
      />
      {bulkEditing && (
        <EgressBulkDomainDialog
          endpoints={catalog.endpoints}
          onClose={() => setBulkEditing(false)}
          onSaved={() => {
            setBulkEditing(false)
            setNotice(t('Domains saved'))
            refresh()
          }}
        />
      )}
      <div className='flex shrink-0 flex-col gap-3'>
        <div className='flex items-center justify-between gap-2'>
          <p className='text-sm font-semibold'>{t('Region groups')}</p>
          <Button size='sm' onClick={() => setCreating(true)}>
            {t('Create region group')}
          </Button>
        </div>
        <EgressGroupsPanel
          groups={catalog.groups}
          endpoints={catalog.endpoints}
          isPending={catalog.isLoading}
          isError={catalog.isError}
          isIncomplete={catalog.isIncomplete}
          loaded={catalog.loaded}
          onRetry={refresh}
          onCreate={() => setCreating(true)}
          onEdit={(group) => {
            groupDialogSeq.current += 1
            setExpectedRevision(undefined)
            setGroupConflict({ status: 'idle' })
            setEditing(group)
          }}
          onDelete={(group) => {
            deleteDialogSeq.current += 1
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
            groupDialogSeq.current += 1
            setCreating(false)
            setEditing(null)
            setExpectedRevision(undefined)
            setGroupConflict({ status: 'idle' })
          }}
          onSaved={() => {
            groupDialogSeq.current += 1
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
            deleteDialogSeq.current += 1
            setDeleting(null)
            setDeletingRevision(undefined)
            setDeleteConflict({ status: 'idle' })
          }}
          onDeleted={() => {
            deleteDialogSeq.current += 1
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

/** Short failure reason for a probe result: code first, HTTP status second. */
function testFailureReason(
  result: EgressEndpointTestResult,
  t: (key: string, options?: Record<string, unknown>) => string
): string {
  if (result.failure_reason) {
    return egressFailureText(
      {
        id: '',
        kind: 'cluster_node',
        source_key: '',
        name: '',
        group_ids: [],
        enabled: true,
        online: false,
        eligible: false,
        unavailable_reason: result.unavailable_reason ?? '',
        relay_url: '',
        exit_ip: null,
        region: null,
        latency_ms: result.latency_ms,
        checked_at: result.checked_at,
        bound_channel_count: 0,
        probe_state: 'failed',
        failure_reason: result.failure_reason,
        failure_detail: result.failure_detail,
      },
      t as never
    )
  }
  if (result.unavailable_reason) {
    return egressFailureText(
      {
        id: '',
        kind: 'cluster_node',
        source_key: '',
        name: '',
        group_ids: [],
        enabled: true,
        online: false,
        eligible: false,
        unavailable_reason: result.unavailable_reason,
        relay_url: '',
        exit_ip: null,
        region: null,
        latency_ms: result.latency_ms,
        checked_at: result.checked_at,
        bound_channel_count: 0,
      },
      t as never
    )
  }
  return t('Probe failed')
}

/** Region group cards: three columns on wide screens, two on tablets. */
export function EgressGroupsPanel(props: {
  groups: EgressGroup[]
  endpoints?: EgressEndpoint[]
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
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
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
      <p className='text-muted-foreground p-2 text-sm'>{t('Loading...')}</p>
    )
  }
  const loaded = props.loaded ?? !props.isIncomplete
  if (props.groups.length === 0 && loaded) {
    return (
      <div className='flex flex-col items-start gap-3 rounded-lg border p-4 text-sm'>
        <p className='text-muted-foreground'>{t('No region groups yet.')}</p>
        <Button size='sm' onClick={props.onCreate}>
          {t('Create region group')}
        </Button>
      </div>
    )
  }
  const endpointsById = new Map(
    (props.endpoints ?? []).map((endpoint) => [endpoint.id, endpoint])
  )
  return (
    <div className='flex flex-col gap-2'>
      {props.isIncomplete && (
        <p className='text-destructive text-xs' role='alert'>
          {t(
            'Egress catalog is incomplete: some nodes or groups were not loaded'
          )}
        </p>
      )}
      {!loaded && props.groups.length === 0 && (
        <p className='text-muted-foreground p-2 text-sm'>
          {t('Egress catalog is not loaded yet')}
        </p>
      )}
      <div className='grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3'>
        {props.groups.map((group) => {
          const onlineCount = egressGroupOnlineCount(
            group,
            props.endpoints ?? []
          )
          // The API reports the available count at load time; a live probe
          // refresh can move it, so the row follows the loaded members and
          // only falls back to the reported count when they are unknown.
          const eligibleCount = group.endpoint_ids.some((id) =>
            endpointsById.has(id)
          )
            ? onlineCount
            : group.eligible_count
          return (
            <article
              key={group.id}
              className='bg-card flex min-w-0 flex-col gap-2 rounded-lg border p-3'
            >
              <div className='flex items-start justify-between gap-2'>
                <div className='min-w-0 space-y-0.5'>
                  <div className='flex flex-wrap items-center gap-1.5'>
                    <span className='truncate text-sm font-semibold'>
                      {group.name}
                    </span>
                    <Badge variant='outline' className='h-5 px-1.5 text-[11px]'>
                      #{group.id}
                    </Badge>
                    {!group.enabled && (
                      <Badge
                        variant='secondary'
                        className='h-5 px-1.5 text-[11px]'
                      >
                        {t('Disabled')}
                      </Badge>
                    )}
                  </div>
                  {group.description && (
                    <p className='text-muted-foreground text-xs break-words'>
                      {group.description}
                    </p>
                  )}
                </div>
                <div className='flex shrink-0 items-center gap-1'>
                  <RowIconActions
                    menuLabel={t('Actions for {{name}}', { name: group.name })}
                    actions={[
                      {
                        id: 'edit',
                        label: t('Edit group {{name}}', { name: group.name }),
                        icon: <Pencil className='size-4' aria-hidden />,
                        onSelect: () => props.onEdit(group),
                      },
                      {
                        id: 'delete',
                        label: t('Delete group {{name}}', {
                          name: group.name,
                        }),
                        icon: <Trash2 className='size-4' aria-hidden />,
                        destructive: true,
                        onSelect: () => props.onDelete(group),
                      },
                    ]}
                  />
                </div>
              </div>
              <dl className='grid grid-cols-2 gap-2 text-xs'>
                <div>
                  <dt className='text-muted-foreground'>{t('Members')}</dt>
                  <dd className='font-mono tabular-nums'>
                    {formatNumber(group.endpoint_ids.length, locale)}
                  </dd>
                </div>
                <div>
                  <dt className='text-muted-foreground'>{t('Online')}</dt>
                  <dd className='font-mono tabular-nums'>
                    {formatNumber(onlineCount, locale)}
                  </dd>
                </div>
              </dl>
              <p className='text-muted-foreground flex flex-wrap gap-x-1 text-xs'>
                <span>
                  {t('{{eligible}} / {{total}} nodes available', {
                    eligible: formatNumber(eligibleCount, locale),
                    total: formatNumber(group.endpoint_ids.length, locale),
                  })}
                </span>
                <span aria-hidden='true'>·</span>
                <span>
                  {t('{{count}} channels bound', {
                    count: formatNumber(group.bound_channel_count, locale),
                  })}
                </span>
              </p>
              <div className='flex flex-wrap items-center gap-1'>
                {group.endpoint_ids.length === 0 ? (
                  <span className='text-muted-foreground text-xs'>-</span>
                ) : (
                  group.endpoint_ids.map((id) => {
                    const endpoint = endpointsById.get(id)
                    const failed =
                      endpoint !== undefined && egressNodeOffline(endpoint)
                    return (
                      <Badge
                        key={id}
                        variant='outline'
                        className='h-5 px-1.5 text-[11px]'
                      >
                        <span
                          className={
                            failed
                              ? 'bg-destructive me-1 size-1.5 rounded-full'
                              : 'me-1 size-1.5 rounded-full bg-emerald-500'
                          }
                          aria-hidden='true'
                        />
                        {endpoint?.name || endpoint?.source_key || `#${id}`}
                      </Badge>
                    )
                  })
                )}
              </div>
            </article>
          )
        })}
      </div>
    </div>
  )
}
